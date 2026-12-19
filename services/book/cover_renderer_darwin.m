//go:build darwin && cgo && !ios

#import <PDFKit/PDFKit.h>
#import <ImageIO/ImageIO.h>

// Each worker owns an independent document. Render directly into a pixel-sized
// bitmap so screen scale and AppKit's current graphics context don't affect it.
int hrRenderCover(const char *path, void **result) {
    @autoreleasepool {
        CGContextRef context = NULL;
        CGImageRef image = NULL;
        CGImageDestinationRef encoder = NULL;
        @try {
            NSString *name = [NSString stringWithUTF8String:path];
            if (!name) return 0;
            NSURL *url = [NSURL fileURLWithPath:name];
            PDFDocument *document = [[[PDFDocument alloc] initWithURL:url] autorelease];
            if (document.isLocked || !document.pageCount) return 0;
            PDFPage *page = [document pageAtIndex:0];
            if (!page.pageRef) return 0;
            NSRect box = [page boundsForBox:kPDFDisplayBoxCropBox];
            BOOL swapped = page.rotation % 180 != 0;
            CGFloat w = swapped ? box.size.height : box.size.width;
            CGFloat h = swapped ? box.size.width : box.size.height;
            if (!isfinite(w) || !isfinite(h) || w <= 0 || h <= 0) return 0;
            CGFloat scale = MIN(260.0 / w, 280.0 / h);
            if (!isfinite(scale) || scale <= 0) return 0;
            size_t width = MIN(260, ceil(w * scale));
            size_t height = MIN(280, ceil(h * scale));
            CGColorSpaceRef rgb = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
            if (!rgb) return 0;
            context = CGBitmapContextCreate(NULL, width, height, 8, 0, rgb, kCGImageAlphaNoneSkipLast);
            CGColorSpaceRelease(rgb);
            if (!context) return 0;
            CGContextSetRGBFillColor(context, 1, 1, 1, 1);
            CGContextFillRect(context, CGRectMake(0, 0, width, height));
            CGContextScaleCTM(context, scale, scale);
            [page drawWithBox:kPDFDisplayBoxCropBox toContext:context];
            image = CGBitmapContextCreateImage(context);
            if (!image) return 0;
            NSMutableData *jpeg = [NSMutableData data];
            encoder = CGImageDestinationCreateWithData((CFMutableDataRef)jpeg, CFSTR("public.jpeg"), 1, NULL);
            if (!encoder) return 0;
            NSDictionary *options = @{(NSString *)kCGImageDestinationLossyCompressionQuality: @0.82};
            CGImageDestinationAddImage(encoder, image, (CFDictionaryRef)options);
            if (!CGImageDestinationFinalize(encoder) || !jpeg.length || jpeg.length > INT_MAX) return 0;
            *result = malloc(jpeg.length);
            if (!*result) return 0;
            memcpy(*result, jpeg.bytes, jpeg.length);
            return (int)jpeg.length;
        } @catch (NSException *exception) {
            // A malformed PDF must not unwind through the Go call frame.
            return 0;
        } @finally {
            if (encoder) CFRelease(encoder);
            if (image) CGImageRelease(image);
            if (context) CGContextRelease(context);
        }
    }
}
