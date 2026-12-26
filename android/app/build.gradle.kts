plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}
android {
    namespace = "app.tether.link"
    compileSdk = 36
    defaultConfig {
        applicationId = "app.tether.link"
        minSdk = 29
        targetSdk = 36
        versionCode = 9
        versionName = "0.9"
    }
    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}
kotlin { compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) } }
dependencies {
    // Google's own scanner screen: reads a QR code without a camera permission.
    implementation("com.google.android.gms:play-services-code-scanner:16.1.0")
}
